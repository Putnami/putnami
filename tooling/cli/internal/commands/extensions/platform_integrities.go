package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/robustio"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// maxParallelPlatformResolutions bounds the registry round-trips one lock
// completion runs at once, across every entry it completes.
const maxParallelPlatformResolutions = 8

// defaultResolveTimeout bounds every registry round-trip of one lock
// completion together: an unreachable registry leaves the platforms it did
// not answer for out of the lock, with a warning, and the write goes on.
const defaultResolveTimeout = 60 * time.Second

// unpublishedPlatformCode is the workspaceWarnings code of a structured
// result that reports a platform the registry serves no archive for.
const unpublishedPlatformCode = "extensions.platform_unpublished"

// unresolvedPlatformCode is the workspaceWarnings code of a structured
// result that reports a platform the registry did not answer for.
const unresolvedPlatformCode = "extensions.platform_unresolved"

// lockPrior is the lock entry an artifact's install replaced.
type lockPrior struct {
	entry lockfile.LockEntry
	had   bool
}

// notePrior records, for an update, the entry the install of name replaced.
func (ops artifactOps) notePrior(name string, prior lockfile.LockEntry, hadPrior bool) {
	if ops.priors != nil {
		ops.priors[name] = lockPrior{entry: prior, had: hadPrior}
	}
}

// platformPlan is one lock entry's completion: the platforms it lacks, and
// those of them the lock recorded before (recorded).
type platformPlan struct {
	name     string
	entry    lockfile.LockEntry
	recorded map[string]bool
	missing  []string
}

// planPlatformIntegrities returns the completion of entry: every platform
// ops.publishedPlatforms names and every platform prior recorded, but the
// host's, that entry lacks. Nil means nothing to resolve.
//
// It never copies a prior digest: digests are bound to (name, version,
// platform), so each missing platform is RE-RESOLVED at entry.Version through
// the registry. The host's own platform is skipped — its digest comes only from
// bytes this process downloaded, hashed and verified. A platform entry already
// records is not asked for again, so a complete lock costs no request.
func planPlatformIntegrities(ops artifactOps, name string, prior lockfile.LockEntry, hadPrior bool, entry lockfile.LockEntry) *platformPlan {
	plan := &platformPlan{name: name, entry: entry, recorded: map[string]bool{}}
	if hadPrior {
		for platform := range prior.Integrities {
			plan.recorded[platform] = true
		}
	}
	wanted := map[string]bool{}
	for platform := range plan.recorded {
		wanted[platform] = true
	}
	for _, platform := range ops.publishedPlatforms {
		wanted[platform] = true
	}
	for platform := range wanted {
		if platform == ops.localPlatform || entry.Integrities[platform] != "" {
			continue
		}
		plan.missing = append(plan.missing, platform)
	}
	if len(plan.missing) == 0 {
		return nil
	}
	// wanted is a map, so fix a deterministic order: repeated runs must record
	// the same map and report the same warnings in the same sequence.
	sort.Strings(plan.missing)
	return plan
}

// completeLockIntegrities records, before a command writes lockFile, the
// digest of every platform the registry publishes in each entry of this kind
// (planPlatformIntegrities). It completes each artifact work installed
// against the entry the lock held before, each artifact an update installed
// against the entry ops.priors names, then every other entry the lock pins,
// which this run left at its version, except one that holds only the legacy
// scalar digest. One write completes the whole lock, whichever artifacts the
// command named; the host's digest of an entry this run did not install stays
// absent until an install of it verifies the bytes.
func completeLockIntegrities(ctx context.Context, lockFile *lockfile.LockFile, work []artifactInstallWork, ops artifactOps, quiet bool) {
	var plans []*platformPlan
	done := map[string]bool{}
	add := func(name string, prior lockfile.LockEntry, hadPrior bool) {
		done[name] = true
		entry, ok := ops.lockGet(lockFile, name)
		if !ok {
			return
		}
		if plan := planPlatformIntegrities(ops, name, prior, hadPrior, entry); plan != nil {
			plans = append(plans, plan)
		}
	}
	for i := range work {
		item := &work[i]
		switch {
		case item.local:
			done[item.name] = true
		case item.err == nil && item.result != nil:
			add(item.name, item.prior, item.hadPrior)
		}
	}
	names := slices.Collect(func(yield func(string) bool) {
		for name := range ops.priors {
			if !yield(name) {
				return
			}
		}
	})
	if ops.lockNames != nil {
		names = append(names, ops.lockNames(lockFile)...)
	}
	sort.Strings(names)
	for _, name := range slices.Compact(names) {
		if done[name] {
			continue
		}
		if prior, ok := ops.priors[name]; ok {
			add(name, prior.entry, prior.had)
			continue
		}
		entry, ok := ops.lockGet(lockFile, name)
		if !ok || entry.Version == "" || entry.IsWorkspaceSource() {
			continue
		}
		// An entry that holds only the legacy scalar digest keeps it: a map
		// would make the writer drop the scalar, the sole digest of the
		// platform that wrote it, and only an install of the entry verifies
		// that platform's bytes again.
		if len(entry.Integrities) == 0 && entry.Integrity != "" {
			done[name] = true
			continue
		}
		add(name, entry, true)
	}
	resolvePlatformPlans(ctx, ops, plans, quiet)
	for _, plan := range plans {
		ops.lockSet(lockFile, plan.name, plan.entry)
	}
}

// resolvePlatformPlans resolves the missing platforms of every plan through
// the registry and records each digest in its plan's entry.
//
// The round-trips are independent, so they run together, at most
// maxParallelPlatformResolutions at once and all within ops.resolveTimeout;
// the digests and warnings are then applied in plan order and platform order,
// so the lock bytes and the warnings do not depend on which answer came first.
//
// It is fail-soft by design. A platform that cannot be resolved at the
// version (no archive for that os/arch, network failure, timeout, no advertised
// integrity) is left out with a warning, which degrades that platform to the
// pre-existing unverified per-worktree install path; failing the command
// instead would break every framework bump. A platform the registry answered
// it serves no archive for, while it answered for another platform of the same
// entry, is remembered in this workspace (ops.unpublished): once the command
// has reported it and saves the record, it is not asked for, nor reported,
// again at that version. When an entry's platforms answer 404 and none answers
// with a digest, one platform the entry records is asked for once more (the
// probe): its answer tells an unpublished platform from a request the registry
// does not serve. quiet sends the warnings to the structured result instead of
// stderr.
func resolvePlatformPlans(ctx context.Context, ops artifactOps, plans []*platformPlan, quiet bool) {
	type job struct {
		plan     *platformPlan
		platform string
		goos     string
		goarch   string
		digest   string
		err      error
		skipped  bool
	}
	var jobs []*job
	for _, plan := range plans {
		for _, platform := range plan.missing {
			j := &job{plan: plan, platform: platform}
			goos, goarch, ok := lockfile.SplitPlatformKey(platform)
			switch {
			case !ok:
				j.err = errors.New("malformed platform key")
			case ops.resolvePlatformIntegrity == nil:
				j.err = errors.New("no cross-platform resolver for this artifact kind")
			case ops.unpublished.has(plan.name, plan.entry.Version, platform):
				j.skipped = true
			default:
				j.goos, j.goarch = goos, goarch
			}
			jobs = append(jobs, j)
		}
	}

	timeout := ops.resolveTimeout
	if timeout <= 0 {
		timeout = defaultResolveTimeout
	}
	resolveCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	slots := make(chan struct{}, maxParallelPlatformResolutions)
	var resolving sync.WaitGroup
	for _, j := range jobs {
		if j.err != nil || j.skipped {
			continue
		}
		resolving.Add(1)
		go func() {
			defer resolving.Done()
			select {
			case slots <- struct{}{}:
			case <-resolveCtx.Done():
				j.err = resolveCtx.Err()
				return
			}
			defer func() { <-slots }()
			j.digest, j.err = ops.resolvePlatformIntegrity(resolveCtx, j.plan.name, j.plan.entry.Version, j.goos, j.goarch)
		}()
	}
	resolving.Wait()

	// A 404 is remembered only when the registry answered this run for
	// another platform of the same entry: it served that version to this
	// request's identity, so the 404 says the platform is not published, not
	// that the request lacked a credential.
	answered := map[*platformPlan]bool{}
	notServed := map[*platformPlan]bool{}
	for _, j := range jobs {
		switch {
		case j.skipped:
		case j.err == nil:
			answered[j.plan] = true
		case errors.Is(j.err, extension.ErrArchiveNotServed):
			notServed[j.plan] = true
		}
	}
	// A plan with a 404 and no answer with a digest probes one platform its
	// entry already records: when the registry serves that one, it serves the
	// version to this request's identity, and the 404s are unambiguous. A lock
	// that records every platform but an unpublished one is then asked for it
	// once, not on every write.
	if ops.unpublished != nil && ops.resolvePlatformIntegrity != nil {
		var probes []*platformPlan
		for _, plan := range plans {
			if notServed[plan] && !answered[plan] && probePlatform(plan) != "" {
				probes = append(probes, plan)
			}
		}
		var probing sync.WaitGroup
		var mu sync.Mutex
		for _, plan := range probes {
			goos, goarch, ok := lockfile.SplitPlatformKey(probePlatform(plan))
			if !ok {
				continue
			}
			probing.Add(1)
			go func() {
				defer probing.Done()
				select {
				case slots <- struct{}{}:
				case <-resolveCtx.Done():
					return
				}
				defer func() { <-slots }()
				if _, err := ops.resolvePlatformIntegrity(resolveCtx, plan.name, plan.entry.Version, goos, goarch); err == nil {
					mu.Lock()
					answered[plan] = true
					mu.Unlock()
				}
			}()
		}
		probing.Wait()
	}
	for _, j := range jobs {
		plan := j.plan
		switch {
		case j.skipped:
		case j.err == nil:
			plan.entry.SetPlatformIntegrity(j.platform, j.digest)
		case errors.Is(j.err, extension.ErrArchiveNotServed) && answered[plan] && ops.unpublished != nil:
			ops.unpublished.add(plan.name, plan.entry.Version, j.platform)
			ops.warnPlatform(quiet, unpublishedPlatformCode, platformWarning(plan, j.platform, j.err)+
				"; it is not asked for again at this version in this workspace")
		case errors.Is(j.err, extension.ErrArchiveNotServed):
			ops.warnPlatform(quiet, unpublishedPlatformCode, platformWarning(plan, j.platform, j.err))
		default:
			ops.warnPlatform(quiet, unresolvedPlatformCode, platformWarning(plan, j.platform, j.err))
		}
	}
}

// platformWarning words a platform a plan's entry is left without.
func platformWarning(plan *platformPlan, platform string, reason error) string {
	if plan.recorded[platform] {
		return fmt.Sprintf("%s: dropping %s from the lock — no integrity at %s: %v", plan.name, platform, plan.entry.Version, reason)
	}
	return fmt.Sprintf("%s: the lock records no %s digest — no integrity at %s: %v", plan.name, platform, plan.entry.Version, reason)
}

// warnPlatform reports message on stderr, or, under a structured command
// (quiet) that collects them, in its result's workspaceWarnings.
func (ops artifactOps) warnPlatform(quiet bool, code, message string) {
	if quiet && ops.notices != nil {
		ops.notices.warn(code, message)
		return
	}
	iox.Fprintf(os.Stderr, "  ! %s\n", message)
}

// unpublishedPlatformsPath is the record of the platforms the registry serves
// no archive for, under the workspace's ignored .putnami directory: it belongs
// to this checkout, is never committed and reaches no cache key.
func unpublishedPlatformsPath(wsRoot string) string {
	return filepath.Join(wsRoot, ".putnami", "registry", "unpublished-platforms.json")
}

// unpublishedPlatforms is the record of the (registry, name, version,
// platform) entries the registry answered it serves no archive for. An entry
// is asked for once: a later version, or another registry, is asked for
// again. Deleting the file asks for every entry again. A nil record remembers
// nothing.
type unpublishedPlatforms struct {
	path     string
	registry string
	loaded   bool
	changed  bool
	triples  map[string]bool
}

// newUnpublishedPlatforms returns the record at path for the registry whose
// redacted URL is registry.
func newUnpublishedPlatforms(path, registry string) *unpublishedPlatforms {
	return &unpublishedPlatforms{path: path, registry: registry}
}

func (u *unpublishedPlatforms) key(name, version, platform string) string {
	return u.registry + " " + name + "@" + version + " " + platform
}

// load reads the record once. An unreadable or malformed record is an empty
// one: the platforms are asked for again.
func (u *unpublishedPlatforms) load() {
	if u.loaded {
		return
	}
	u.loaded = true
	u.triples = map[string]bool{}
	data, err := os.ReadFile(u.path)
	if err != nil {
		return
	}
	var keys []string
	if json.Unmarshal(data, &keys) != nil {
		return
	}
	for _, key := range keys {
		u.triples[key] = true
	}
}

func (u *unpublishedPlatforms) has(name, version, platform string) bool {
	if u == nil {
		return false
	}
	u.load()
	return u.triples[u.key(name, version, platform)]
}

func (u *unpublishedPlatforms) add(name, version, platform string) {
	if u == nil {
		return
	}
	u.load()
	key := u.key(name, version, platform)
	if !u.triples[key] {
		u.triples[key] = true
		u.changed = true
	}
}

// save writes the record when it changed. A command saves it once it
// succeeded, so a platform whose warning a failed command could not report is
// asked for, and reported, again. A failed write means the same.
func (u *unpublishedPlatforms) save() {
	if u == nil || !u.changed {
		return
	}
	keys := make([]string, 0, len(u.triples))
	for key := range u.triples {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(u.path), 0o755) != nil {
		return
	}
	if robustio.WriteFile(u.path, append(data, '\n'), 0o644, nil) == nil {
		u.changed = false
	}
}

// probePlatform is the platform whose answer tells whether the registry
// serves a plan's version to this request: the first, in order, that the
// entry records. "" when it records none.
func probePlatform(plan *platformPlan) string {
	platforms := make([]string, 0, len(plan.entry.Integrities))
	for platform, digest := range plan.entry.Integrities {
		if digest != "" {
			platforms = append(platforms, platform)
		}
	}
	if len(platforms) == 0 {
		return ""
	}
	sort.Strings(platforms)
	return platforms[0]
}
