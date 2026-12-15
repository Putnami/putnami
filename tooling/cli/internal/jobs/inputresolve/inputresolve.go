// Package inputresolve expands the input selectors a run reads: it asks the
// extension that lists a selector in runtime.inputSelectors, through the
// workspace protocol's input-resolve call, and keeps each answer for the
// length of the process, and in a record for the next runs, while the digest
// of its basis holds.
//
// The core knows no selector. An extension answers which files a selector
// reads in a project and the basis it computed them from
// (wsproto.InputBasis); the resolver checks the answer against the request,
// hashes the tree as the basis selects it (wsproto.InputBasisDigestFrom, each
// file's bytes answered through the machine-local file index), and asks again
// for one input when that digest changes. An error answer, a failed call
// and a rejected answer fail the input (store.ErrInputSelector), and none is
// kept.
package inputresolve

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// provider answers one input-resolve request for one extension.
// workspace.ExecProbeProvider is the production provider.
type provider interface {
	ResolveInputs(wsproto.InputResolveRequest) (wsproto.InputResolveResult, error)
}

// Resolver answers input queries for a set of extensions. It is safe for
// concurrent use: answers are kept under one lock, and the calls to one
// extension run one at a time, so one extension process answers one request
// at a time and a query that waits for a call reads its answer.
type Resolver struct {
	root string
	// listed maps an extension's name to the selectors its manifest lists.
	listed map[string][]string
	// newProvider builds an extension's provider on its first call.
	newProvider func(name string) provider

	// records are the answers kept between runs; nil keeps none.
	records *records

	mu        sync.Mutex
	providers map[string]provider
	answers   map[string]kept
	calls     map[string]*sync.Mutex
}

// kept is one answer the resolver keeps, with the digest of its basis when it
// was received.
type kept struct {
	expansion store.InputExpansion
	digest    string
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
	resolver := newResolver(ws.Root, extensions, func(name string) provider {
		ext := byName[name]
		return &workspace.ExecProbeProvider{
			Extension:         ext.Name,
			Dir:               ws.Root,
			Context:           ctx,
			Resolve:           runtimeResolver(ctx, ws, ext, report),
			PreparedBeforeRun: !extension.StartsRepositoryCode(ws.Root, ext),
		}
	})
	resolver.records = newRecords(store.ResolveArtifactStoreRoot(ws.Root), ws.Root, byName, ws.ProbeDigest)
	return resolver
}

// newResolver is New with the provider of each extension built by
// newProvider.
func newResolver(root string, extensions []*extensionmodel.ExtensionDescription, newProvider func(string) provider) *Resolver {
	listed := make(map[string][]string, len(extensions))
	for _, ext := range extensions {
		if ext == nil {
			continue
		}
		if _, known := listed[ext.Name]; known {
			continue
		}
		listed[ext.Name] = nil
		if ext.Runtime != nil {
			listed[ext.Name] = slices.Clone(ext.Runtime.InputSelectors)
		}
	}
	return &Resolver{
		root:        root,
		listed:      listed,
		newProvider: newProvider,
		providers:   make(map[string]provider),
		answers:     make(map[string]kept),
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

// ResolveInput answers one query: the answer the resolver keeps when the
// digest of its basis holds, or the extension's answer to a request for this
// input alone. Every failure wraps store.ErrInputSelector, and a nil resolver
// fails every query.
func (r *Resolver) ResolveInput(query store.InputQuery) (store.InputExpansion, error) {
	if r == nil {
		return store.InputExpansion{}, fmt.Errorf("%w: no resolver expands selector %q", store.ErrInputSelector, query.Selector)
	}
	asked, err := r.request(query)
	if err != nil {
		return store.InputExpansion{}, err
	}
	key := answerKey(query.Extension, asked)
	if expansion, ok := r.exact(key, query.Dir); ok {
		return expansion, nil
	}
	call := r.call(query.Extension)
	call.Lock()
	defer call.Unlock()
	// A call that held the lock may have answered this input.
	if expansion, ok := r.exact(key, query.Dir); ok {
		return expansion, nil
	}
	if expansion, ok := r.recorded(query.Extension, key, query.Dir); ok {
		return expansion, nil
	}
	// An answer that lists a file removed before its basis is digested is
	// stale: ask again, and keep the last answer whatever it lists.
	for attempt := 1; ; attempt++ {
		answers, err := r.ask(query.Extension, []wsproto.InputResolveQuery{asked})
		if err != nil {
			return store.InputExpansion{}, fmt.Errorf("%w: %s %s: %w", store.ErrInputSelector, query.Extension, query.Selector, err)
		}
		answer := answers[0]
		if answer.Error != "" {
			return store.InputExpansion{}, fmt.Errorf("%w: %s answers %s in %s: %s",
				store.ErrInputSelector, query.Extension, query.Selector, asked.Project, answer.Error)
		}
		expansion, recorded, err := r.keep(query.Extension, key, query.Dir, answer, attempt == staleAnswerAsks)
		if err != nil {
			return store.InputExpansion{}, fmt.Errorf("%w: %s %s in %s: %w", store.ErrInputSelector, query.Extension, query.Selector, asked.Project, err)
		}
		if recorded {
			return expansion, nil
		}
	}
}

// PrimeInputs asks each extension once, in one request, for every query it
// keeps no answer for, and keeps each answer that is not an error and lists
// no file that is gone. A nil resolver asks nothing. An answer
// it keeps is checked when ResolveInput reads it. A query the resolver
// refuses, an error answer, an answer it did not keep and a failed call are
// left to ResolveInput, which reports them for the input that reads them.
func (r *Resolver) PrimeInputs(queries []store.InputQuery) {
	if r == nil {
		return
	}
	byExtension := make(map[string][]pendingInput)
	seen := make(map[string]bool)
	for _, query := range queries {
		asked, err := r.request(query)
		if err != nil {
			continue
		}
		key := answerKey(query.Extension, asked)
		if seen[key] || r.holds(key) {
			continue
		}
		seen[key] = true
		byExtension[query.Extension] = append(byExtension[query.Extension], pendingInput{asked: asked, dir: query.Dir, key: key})
	}
	names := make([]string, 0, len(byExtension))
	for name := range byExtension {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r.prime(name, byExtension[name])
	}
}

// pendingInput is one input PrimeInputs asks for: the query, its project
// directory and the key its answer is kept at.
type pendingInput struct {
	asked wsproto.InputResolveQuery
	dir   string
	key   string
}

// prime asks one extension, in one request, for each of inputs it keeps no
// answer for once its call lock is held.
func (r *Resolver) prime(name string, inputs []pendingInput) {
	call := r.call(name)
	call.Lock()
	defer call.Unlock()
	var ask []pendingInput
	for _, input := range inputs {
		if r.holds(input.key) {
			continue
		}
		if _, ok := r.recorded(name, input.key, input.dir); ok {
			continue
		}
		ask = append(ask, input)
	}
	if len(ask) == 0 {
		return
	}
	asked := make([]wsproto.InputResolveQuery, len(ask))
	for i, input := range ask {
		asked[i] = input.asked
	}
	answers, err := r.ask(name, asked)
	if err != nil {
		return
	}
	for i, answer := range answers {
		if answer.Error == "" {
			_, _, _ = r.keep(name, ask[i].key, ask[i].dir, answer, false)
		}
	}
}

// holds reports whether the resolver keeps an answer at key.
func (r *Resolver) holds(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.answers[key]
	return ok
}

// SelectsInput reports whether the expansion of a query reads rel, a slash
// path relative to the query's directory: a file it lists, or a path a set of
// its basis selects, so a path that a write removed or created is still
// answered. A set selects a file wsproto.IsNamedOnlyInput reports only when it
// names that file (wsproto.SelectsPath); a listed file is read whatever its
// name. A query the resolver cannot answer selects every path but such a file:
// the extension reads one only when it lists it, and a failed answer lists
// nothing.
func (r *Resolver) SelectsInput(query store.InputQuery, rel string) bool {
	expansion, err := r.ResolveInput(query)
	return expansionSelects(expansion, err, rel)
}

// expansionSelects is SelectsInput for the outcome of one resolution.
func expansionSelects(expansion store.InputExpansion, err error, rel string) bool {
	if err != nil {
		return !wsproto.IsNamedOnlyInput(rel)
	}
	if _, found := slices.BinarySearch(expansion.Files, rel); found {
		return true
	}
	return basisSelects(expansion.Basis, rel)
}

// basisSelects reports whether a set of either kind of basis selects rel.
func basisSelects(basis wsproto.InputBasis, rel string) bool {
	for _, sets := range [][][]string{basis.Content, basis.Listing} {
		for _, set := range sets {
			if wsproto.SelectsPath(rel, set) {
				return true
			}
		}
	}
	return false
}

// request turns a query into the input the resolver asks for, or refuses it:
// an extension that does not list the selector, and a directory outside the
// workspace root.
func (r *Resolver) request(query store.InputQuery) (wsproto.InputResolveQuery, error) {
	if !slices.Contains(r.listed[query.Extension], query.Selector) {
		return wsproto.InputResolveQuery{}, fmt.Errorf("%w: extension %s does not list selector %q in runtime.inputSelectors",
			store.ErrInputSelector, query.Extension, query.Selector)
	}
	rel, err := filepath.Rel(r.root, query.Dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return wsproto.InputResolveQuery{}, fmt.Errorf("%w: project directory %s is outside the workspace %s",
			store.ErrInputSelector, query.Dir, r.root)
	}
	return wsproto.InputResolveQuery{
		Project:  filepath.ToSlash(rel),
		Selector: query.Selector,
		Patterns: slices.Clone(query.Patterns),
	}, nil
}

// answerKey identifies an input by its extension, project, selector and
// pattern set, whose order and repeats carry no meaning.
func answerKey(extensionName string, asked wsproto.InputResolveQuery) string {
	patterns := slices.Clone(asked.Patterns)
	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	return extensionName + "\x00" + asked.Project + "\x00" + asked.Selector + "\x00" + strings.Join(patterns, "\x00")
}

// exact returns the answer kept at key while the digest of its basis under dir
// holds. An answer whose digest moved, or cannot be computed, is dropped.
func (r *Resolver) exact(key, dir string) (store.InputExpansion, bool) {
	r.mu.Lock()
	answer, ok := r.answers[key]
	r.mu.Unlock()
	if !ok {
		return store.InputExpansion{}, false
	}
	digest, err := basisDigest(dir, answer.expansion.Basis)
	if err == nil && digest == answer.digest {
		return answer.expansion, true
	}
	r.mu.Lock()
	if current, ok := r.answers[key]; ok && current.digest == answer.digest {
		delete(r.answers, key)
	}
	r.mu.Unlock()
	return store.InputExpansion{}, false
}

// basisDigest is wsproto.InputBasisDigest of the tree under dir as basis
// selects it, with each selected file's bytes answered through the
// machine-local file index (internal/fileindex): a file whose stat is the
// one recorded with its raw SHA-256 is not read
// again. The digest is the protocol's, so a kept answer holds exactly while
// the protocol's digest does.
func basisDigest(dir string, basis wsproto.InputBasis) (string, error) {
	return wsproto.InputBasisDigestFrom(dir, basis, indexedFileDigest)
}

// indexedFileDigest is the raw SHA-256 of the file at abs, read through the
// file index under the raw-content reading every input hash shares.
func indexedFileDigest(abs string) ([]byte, error) {
	return fileindex.Digest(abs, fileindex.RawContent, func() ([]byte, error) {
		file, err := os.Open(abs) //nolint:gosec // a path the basis walk listed under the project directory
		if err != nil {
			return nil, err
		}
		defer file.Close() //nolint:errcheck // read-only handle
		h := sha256.New()
		if _, err := io.Copy(h, file); err != nil {
			return nil, err
		}
		return h.Sum(nil), nil
	})
}

// staleAnswerAsks bounds how many times ResolveInput asks for one input while
// each answer lists a file that is gone once its basis is digested.
const staleAnswerAsks = 3

// recorded returns the answer the records hold for key, and keeps it, when
// the digest of its basis under dir holds and every file it lists is there.
func (r *Resolver) recorded(extensionName, key, dir string) (store.InputExpansion, bool) {
	answer, ok := r.records.read(extensionName, key)
	if !ok {
		return store.InputExpansion{}, false
	}
	digest, err := basisDigest(dir, answer.expansion.Basis)
	if err != nil || digest != answer.digest {
		return store.InputExpansion{}, false
	}
	for _, rel := range answer.expansion.Files {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			return store.InputExpansion{}, false
		}
	}
	r.mu.Lock()
	r.answers[key] = answer
	r.mu.Unlock()
	return answer.expansion, true
}

// keep records an answer that is not an error at key with the digest of its
// basis under dir, in the resolver and in the records of extensionName, and
// returns it as an expansion, with whether it recorded it.
//
// The digest reads the tree after the extension listed it. A listed file that
// is gone by then was removed in between, as a write through a temporary file
// and a rename removes one, so the digest describes a tree the list does not.
// Such an answer is recorded only with evenStale: the extension then lists a
// file that stays missing, and the key that reads the answer reports it. A
// path of the basis that is gone when the digest reads it makes the answer
// stale alike, and an error once evenStale.
func (r *Resolver) keep(extensionName, key, dir string, answer wsproto.InputResolveAnswer, evenStale bool) (store.InputExpansion, bool, error) {
	expansion := store.InputExpansion{Files: slices.Clone(answer.Files), Basis: answer.Basis}
	digest, err := basisDigest(dir, answer.Basis)
	if err != nil {
		// A path the walk listed and that is gone when it reads it was
		// removed in between: the answer is stale for the same reason.
		if !evenStale && errors.Is(err, fs.ErrNotExist) {
			return expansion, false, nil
		}
		return store.InputExpansion{}, false, fmt.Errorf("digest the answer's basis: %w", err)
	}
	if !evenStale {
		for _, rel := range expansion.Files {
			if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); errors.Is(err, os.ErrNotExist) {
				return expansion, false, nil
			}
		}
	}
	r.mu.Lock()
	r.answers[key] = kept{expansion: expansion, digest: digest}
	r.mu.Unlock()
	r.records.write(extensionName, key, kept{expansion: expansion, digest: digest})
	return expansion, true, nil
}

// call returns the lock that runs the calls to one extension one at a time.
func (r *Resolver) call(name string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	call, ok := r.calls[name]
	if !ok {
		call = &sync.Mutex{}
		r.calls[name] = call
	}
	return call
}

// ask sends one request to an extension and returns its answers in request
// order. The caller holds the extension's call lock.
func (r *Resolver) ask(name string, inputs []wsproto.InputResolveQuery) ([]wsproto.InputResolveAnswer, error) {
	r.mu.Lock()
	p, ok := r.providers[name]
	if !ok {
		p = r.newProvider(name)
		r.providers[name] = p
	}
	r.mu.Unlock()
	result, err := p.ResolveInputs(wsproto.InputResolveRequest{
		Version:   wsproto.InputResolveProtocolVersion,
		Extension: name,
		Inputs:    inputs,
	})
	if err != nil {
		return nil, err
	}
	if len(result.Inputs) != len(inputs) {
		return nil, errors.New("the answer does not answer every asked input")
	}
	return result.Inputs, nil
}

// Matcher returns the resolver as the selector matcher change impact reads
// (workspace.InputSelectorMatcher). A nil resolver's matcher selects every
// path for each selector.
//
// The matcher resolves each query once (ResolveInput) and answers every later
// path from that expansion. Change impact asks the same query for each changed
// path of a project and each task that declares the selector, and each
// ResolveInput digests the answer's basis again. A
// selection writes nothing in the work tree, so the expansion one resolution checked
// is the one each later resolution would check again; keys, which the run
// computes after the selection, read the resolver directly and check their
// expansion as before. A matcher therefore lives as long as one selection.
func (r *Resolver) Matcher() workspace.InputSelectorMatcher {
	return &matcher{r: r, resolved: make(map[resolvedQuery]store.InputExpansion)}
}

// matcher adapts a Resolver to workspace.InputSelectorMatcher, resolving each
// query once. A resolution that fails is not kept: the next path asks again,
// as the resolver does.
type matcher struct {
	r *Resolver

	mu       sync.Mutex
	resolved map[resolvedQuery]store.InputExpansion
}

// resolvedQuery names one query a matcher resolved: the answer's key and the
// project directory its basis is digested under.
type resolvedQuery struct {
	key string
	dir string
}

func (m *matcher) SelectsInput(query workspace.InputSelectorQuery, rel string) bool {
	converted := store.InputQuery(query)
	if m.r == nil {
		return m.r.SelectsInput(converted, rel)
	}
	asked, err := m.r.request(converted)
	if err != nil {
		return m.r.SelectsInput(converted, rel)
	}
	id := resolvedQuery{key: answerKey(converted.Extension, asked), dir: converted.Dir}
	m.mu.Lock()
	expansion, ok := m.resolved[id]
	m.mu.Unlock()
	if !ok {
		expansion, err = m.r.ResolveInput(converted)
		if err == nil {
			m.mu.Lock()
			m.resolved[id] = expansion
			m.mu.Unlock()
		}
	}
	return expansionSelects(expansion, err, rel)
}

func (m *matcher) PrimeInputs(queries []workspace.InputSelectorQuery) {
	converted := make([]store.InputQuery, len(queries))
	for i, query := range queries {
		converted[i] = store.InputQuery(query)
	}
	m.r.PrimeInputs(converted)
}

// AnswerIdentity names what an answer of extensionName depends on beside its
// basis: the protocol version, the implementation identity of the extension
// and the workspace's probe digest, the identity its kept answers are
// recorded under (records). It is "" when answers are not kept: no records,
// or an extension with no implementation identity. The input record keys a
// selector's digest with it.
func (r *Resolver) AnswerIdentity(extensionName string) string {
	if r == nil || r.records == nil {
		return ""
	}
	identity := r.records.identity(extensionName)
	if identity == "" {
		return ""
	}
	return strconv.Itoa(wsproto.InputResolveProtocolVersion) + "\x00" + identity + "\x00" + r.records.probeDigest()
}
