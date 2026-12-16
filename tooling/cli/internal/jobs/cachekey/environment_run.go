package cachekey

import (
	"hash/maphash"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

// The environment identities of one run. A run keys every task, and the
// identity of a task's environment is, but for its project's options, the
// same for every task of an extension, while computing it resolves every
// PATH program the catalog names, reads every machine file and classes every
// variable of the environment. The run computes it once for each distinct
// input (identityInputs) and reuses it for every task that has that input:
// in the key, in the record a run leaves for a held answer, and in the held
// answer's check of that record.
//
// It is held by the run's cache manager (store.CacheManager.Value), never
// longer: a machine process starts each run with a new manager, so a run sees
// a PATH, a machine file or a machine variable that changed since the last.

// runEnvironmentValue is the name of the run's environment identities among
// the cache manager's values.
const runEnvironmentValue = "environment-identities"

// runEnvironment is what a run computed of its tasks' environments.
type runEnvironment struct {
	seed maphash.Seed

	mu sync.Mutex
	// identities are the identities computed, by extension and digest of
	// their inputs; the inputs are compared whole, so two inputs that share
	// a digest never share an identity.
	identities map[identityBucket][]*identityEntry
	// pathTools are the PATH programs resolved, by name and PATH.
	pathTools map[[2]string]string
	// admitted are the inherited entries closed jobs admit, by what the
	// admission reads (admittedInherited).
	admitted map[admissionKey]admission
	// catalogs are the catalog digests computed.
	catalogs map[*extensionproto.EnvironmentCatalog]string

	executableOnce sync.Once
	executableDir  string

	// computed counts the identities computed, for the tests that check the
	// work does not grow with the number of tasks.
	computed atomic.Int64
	// resolved counts the PATH programs resolved, for the same tests.
	resolved atomic.Int64
}

type identityBucket struct {
	ext    *extensionmodel.ExtensionDescription
	digest uint64
}

type identityEntry struct {
	in       identityInputs
	once     sync.Once
	identity string
	err      error
}

// runEnvironmentOf returns the environment identities of the run of cache, or
// nil when there is no cache manager: then every identity is computed.
func runEnvironmentOf(cache *store.CacheManager) *runEnvironment {
	if cache == nil {
		return nil
	}
	run, _ := cache.Value(runEnvironmentValue, func() any {
		return &runEnvironment{
			seed:       maphash.MakeSeed(),
			identities: map[identityBucket][]*identityEntry{},
			pathTools:  map[[2]string]string{},
			admitted:   map[admissionKey]admission{},
			catalogs:   map[*extensionproto.EnvironmentCatalog]string{},
		}
	}).(*runEnvironment)
	return run
}

// RunJobEnvironment returns job's base environment (JobBaseEnv) and its
// environment identity (EnvironmentIdentity) in the run of cache: the
// identity is computed once for the run's tasks whose inputs are equal, and
// the key, the record a run leaves for a held answer and the held answer's
// check of it each read it from there.
func RunJobEnvironment(cache *store.CacheManager, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) ([]string, string, error) {
	run := runEnvironmentOf(cache)
	if run == nil {
		env := JobBaseEnv(ws, job)
		identity, err := EnvironmentIdentity(ws, job, env)
		return env, identity, err
	}
	env := run.jobBaseEnv(ws, job)
	identity, err := run.environmentIdentity(ws, job, env)
	return env, identity, err
}

// environmentIdentity is EnvironmentIdentity, computed once per distinct
// input in the run.
func (r *runEnvironment) environmentIdentity(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, env []string) (string, error) {
	in, ok, err := gatherIdentityInputs(ws, job, env)
	if err != nil || !ok {
		return "", err
	}
	bucket := identityBucket{ext: in.ext, digest: in.digest(r.seed)}
	r.mu.Lock()
	var entry *identityEntry
	for _, candidate := range r.identities[bucket] {
		if candidate.in.equal(in) {
			entry = candidate
			break
		}
	}
	if entry == nil {
		entry = &identityEntry{in: in}
		r.identities[bucket] = append(r.identities[bucket], entry)
	}
	r.mu.Unlock()
	entry.once.Do(func() {
		r.computed.Add(1)
		entry.identity, entry.err = in.identity(r)
	})
	return entry.identity, entry.err
}

// jobBaseEnv is JobBaseEnv, reading this process's executable once per run.
func (r *runEnvironment) jobBaseEnv(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	r.executableOnce.Do(func() {
		if executable, err := os.Executable(); err == nil && executable != "" {
			r.executableDir = filepath.Dir(executable)
		}
	})
	return jobBaseEnv(r, ws, job, r.executableDir)
}

// admittedInherited is toolchain.AdmittedInherited, once per run for the
// jobs that admit the same names of the same inherited environment. A nil
// run filters on every call.
func (r *runEnvironment) admittedInherited(job *jobmodel.ScheduledJob, inherited, declared []string) []string {
	if r == nil {
		return toolchain.AdmittedInherited(job, inherited, declared)
	}
	catalog, network, envInputs := toolchain.ClosedAdmission(job)
	key := admissionKey{catalog: catalog, network: network, envInputs: strings.Join(envInputs, "\x00"), declared: strings.Join(declared, "\x00")}
	r.mu.Lock()
	known, ok := r.admitted[key]
	r.mu.Unlock()
	if ok && slices.Equal(known.inherited, inherited) {
		return known.admitted
	}
	admitted := toolchain.AdmittedInherited(job, inherited, declared)
	r.mu.Lock()
	r.admitted[key] = admission{inherited: inherited, admitted: admitted}
	r.mu.Unlock()
	return admitted
}

// admissionKey is what toolchain.AdmittedInherited reads of a job, its
// project and its task.
type admissionKey struct {
	catalog             *extensionproto.EnvironmentCatalog
	network             bool
	envInputs, declared string
}

// admission is the inherited environment one admission filtered, and what it
// admitted of it.
type admission struct {
	inherited, admitted []string
}

// resolvePathTool is resolvePathTool, once per run for a name and a PATH. A
// nil run resolves on every call.
func (r *runEnvironment) resolvePathTool(name, pathList string) string {
	if r == nil {
		return resolvePathTool(name, pathList)
	}
	key := [2]string{name, pathList}
	r.mu.Lock()
	resolved, ok := r.pathTools[key]
	r.mu.Unlock()
	if ok {
		return resolved
	}
	resolved = resolvePathTool(name, pathList)
	r.resolved.Add(1)
	r.mu.Lock()
	r.pathTools[key] = resolved
	r.mu.Unlock()
	return resolved
}

// catalogDigest is extensionproto.EnvironmentCatalogDigest, once per run for
// a catalog. A nil run digests on every call.
func (r *runEnvironment) catalogDigest(catalog *extensionproto.EnvironmentCatalog) string {
	if r == nil || catalog == nil {
		return extensionproto.EnvironmentCatalogDigest(catalog)
	}
	r.mu.Lock()
	digest, ok := r.catalogs[catalog]
	r.mu.Unlock()
	if ok {
		return digest
	}
	digest = extensionproto.EnvironmentCatalogDigest(catalog)
	r.mu.Lock()
	r.catalogs[catalog] = digest
	r.mu.Unlock()
	return digest
}

// digest returns a digest of in for the run's map, under seed; in.ext is
// the bucket's other half.
func (in identityInputs) digest(seed maphash.Seed) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	field := func(s string) {
		h.WriteString(s)
		h.WriteByte(0)
	}
	list := func(values []string) {
		for _, v := range values {
			field(v)
		}
		h.WriteByte(1)
	}
	field(in.root)
	list(in.settings)
	list(in.registries)
	list(in.entries)
	list(in.capabilities)
	for _, name := range in.settings {
		field(in.configured[name])
	}
	h.WriteByte(1)
	list(in.env)
	list(in.inherited)
	return h.Sum64()
}

// equal reports whether in and other are the same inputs.
func (in identityInputs) equal(other identityInputs) bool {
	return in.ext == other.ext && in.root == other.root &&
		slices.Equal(in.settings, other.settings) && slices.Equal(in.registries, other.registries) &&
		slices.Equal(in.entries, other.entries) && slices.Equal(in.capabilities, other.capabilities) &&
		maps.Equal(in.configured, other.configured) &&
		slices.Equal(in.env, other.env) && slices.Equal(in.inherited, other.inherited)
}
