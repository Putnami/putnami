package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A job whose cache is off by its own contract publishes no key. A cacheable
// job that waits for one still folds what that job stands for,
// or a test that waits for a build a monorepo tool runs keeps one key while
// the build's sources change, and replays a stored result against a rebuilt
// dependency:
//
//   - a keyless dependency in another project contributes its identity: the
//     key it would have, computed from its declared inputs and from its own
//     dependencies, every keyless one of them folded the same way;
//   - a keyless dependency in the job's own project contributes the digest of
//     what reaches it from other projects (KeylessResolver.through): the keys
//     its dependencies publish and the identities of its keyless dependencies
//     in other projects, through its keyless dependencies of the same
//     project. Its own project's files are left out: the job's key reads them
//     already, and a keyless fixer that rewrites them would move the key
//     between a run and the next.
//
// On an edge where a keyless job binds outputs of its dependency as artifact
// inputs, what it relays is the published digest of each output it binds,
// not the dependency's key, as its identity folds them (artifactInputFolds).
// An edge that binds no artifact, or one whose digests are not all
// published, relays what it relays without the binding. An edge to a
// producer that runs without its key relays nothing: the key reading it
// fails with store.ErrUnmanagedGitInput, and its job runs without its key.
//
// An identity never addresses a lookup, a restore or a store. A plan where no
// cacheable job waits for a keyless one computes none.

// KeylessResolver answers what a job's key reads of its dependencies: the
// keys they publish, and for each keyless one, what it stands for.
type KeylessResolver struct {
	// ByKey indexes the plan by job key.
	ByKey map[string]*jobmodel.ScheduledJob
	// Published answers the key a dependency published, when it did.
	Published func(key string) (string, bool)
	// Identity answers the identity of the keyless job at key, false when
	// key names no keyless job whose identity a key reads, and the error
	// that stopped its computation when it could not be computed.
	Identity func(key string) (string, bool, error)
	// WithoutKey reports whether the cacheable job at key ran, or will run,
	// without its key, because Git manages no root its key reads
	// (RunsWithoutKey). Nil when none does.
	WithoutKey func(key string) bool
}

// withoutKey is the error of a key that reads the key of the cacheable job at
// key, which has none: the job reading it runs without its key too, rather
// than key on less than it reads.
func (r KeylessResolver) withoutKey(key string) error {
	if r.WithoutKey == nil || !r.WithoutKey(key) {
		return nil
	}
	return fmt.Errorf("%w: %s, whose key this key reads, runs without its key", store.ErrUnmanagedGitInput, key)
}

// View is the map job's key reads its dependencies' keys from
// (ComputeJobCacheHash): each published key of CacheKeyDependencies, then for
// each keyless dependency what it stands for, and each artifact digest that
// its artifact inputs, and those of the invocation producers its key folds,
// read (artifactDigestKeys) that was published. A keyless job folds the
// identity of each keyless dependency, whatever its project, so its own
// identity covers the whole chain.
//
// A keyless dependency whose identity cannot be computed is the view's
// error: a key that left it out would serve a result produced against
// another dependency. So is a cacheable dependency that runs without its key
// (WithoutKey), directly or through a keyless job of job's own project: the
// error wraps store.ErrUnmanagedGitInput, and job runs without its key too.
func (r KeylessResolver) View(job *jobmodel.ScheduledJob) (map[string]string, error) {
	view := make(map[string]string)
	for _, key := range artifactDigestKeys(job) {
		if value, ok := r.Published(key); ok {
			view[key] = value
		}
	}
	for _, key := range CacheKeyDependencies(job) {
		if value, ok := r.Published(key); ok {
			view[key] = value
			continue
		}
		dependency := r.ByKey[key]
		if dependency == nil {
			continue
		}
		if jobmodel.CanUseCache(dependency) {
			if err := r.withoutKey(key); err != nil {
				return nil, err
			}
			continue
		}
		if !jobmodel.CanUseCache(job) || !sameProject(job, dependency) {
			identity, ok, err := r.Identity(key)
			if err != nil {
				return nil, keylessIdentityError(key, err)
			}
			if ok {
				view[key] = identity
			}
			continue
		}
		digest, err := r.through(job, dependency, map[string]bool{})
		if err != nil {
			return nil, err
		}
		if digest != "" {
			view[key] = digest
		}
	}
	return view, nil
}

// keylessIdentityError is the error of a key that reads the identity of the
// keyless job at key, which err stopped.
func keylessIdentityError(key string, err error) error {
	return fmt.Errorf("the identity of %s, which the key reads: %w", key, err)
}

// through digests what reaches the keyless dependency of job's own project
// from other projects: each key its dependencies publish, or the digests of
// the outputs it binds of one (artifactRelay), and each keyless dependency's
// identity in another project, or what reaches a keyless one of the same
// project in turn. Empty when nothing does. An identity that cannot be
// computed is its error, and so is a dependency that runs without its key
// (withoutKey), checked before any relay.
func (r KeylessResolver) through(job, dependency *jobmodel.ScheduledJob, seen map[string]bool) (string, error) {
	var parts []string
	if err := r.walkThrough(job, dependency, seen, &parts); err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return "", nil
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte("keyless-through-v1\n" + strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

func (r KeylessResolver) walkThrough(job, dependency *jobmodel.ScheduledJob, seen map[string]bool, parts *[]string) error {
	if seen[dependency.Key()] {
		return nil
	}
	seen[dependency.Key()] = true
	// The edges CacheKeyDependencies names, each with the job that declares it.
	for owner := dependency; owner != nil; owner = owner.InvocationProducer {
		for _, key := range owner.DependsOn {
			// A producer that runs without its key keys nothing its outputs
			// relay either: the prediction has no digest of them.
			if err := r.withoutKey(key); err != nil {
				return err
			}
			if relayed, ok := r.artifactRelay(owner, key); ok {
				*parts = append(*parts, relayed...)
				continue
			}
			if value, ok := r.Published(key); ok {
				*parts = append(*parts, key+"="+value)
				continue
			}
			upstream := r.ByKey[key]
			if upstream == nil {
				continue
			}
			if jobmodel.CanUseCache(upstream) {
				continue
			}
			if sameProject(job, upstream) {
				if err := r.walkThrough(job, upstream, seen, parts); err != nil {
					return err
				}
				continue
			}
			identity, ok, err := r.Identity(key)
			if err != nil {
				return keylessIdentityError(key, err)
			}
			if ok {
				*parts = append(*parts, key+"="+identity)
			}
		}
	}
	return nil
}

// artifactRelay returns what owner relays on its edge to the producer at
// key when owner binds outputs of that producer as artifact inputs: the
// published digest of each one, at its ArtifactDigestKey. It reports false
// when owner binds no output of the producer, or when a digest it binds is
// not published: the edge then relays what an edge without a binding relays.
func (r KeylessResolver) artifactRelay(owner *jobmodel.ScheduledJob, key string) ([]string, bool) {
	var parts []string
	for _, input := range owner.ArtifactInputs {
		for _, producer := range input.Producers {
			if producer.Key != key {
				continue
			}
			entry := ArtifactDigestKey(key, input.Output)
			digest, ok := r.Published(entry)
			if !ok {
				return nil, false
			}
			parts = append(parts, entry+"="+digest)
		}
	}
	return parts, len(parts) > 0
}

// KeylessIdentities names the keyless jobs whose identity some cacheable
// job's key reads through a KeylessResolver: each keyless dependency of such
// a job in another project, each one in another project reached through its
// keyless dependencies of its own project, and every keyless dependency of
// those, whose identities theirs fold.
func KeylessIdentities(planned []*jobmodel.ScheduledJob) map[string]bool {
	byKey := JobsByKey(planned)
	needed := make(map[string]bool)
	var mark func(key string)
	mark = func(key string) {
		job := byKey[key]
		if needed[key] || job == nil || jobmodel.CanUseCache(job) {
			return
		}
		needed[key] = true
		for _, dependency := range CacheKeyDependencies(job) {
			mark(dependency)
		}
	}
	for _, job := range planned {
		if job == nil || !jobmodel.CanUseCache(job) {
			continue
		}
		seen := make(map[string]bool)
		var visit func(from *jobmodel.ScheduledJob)
		visit = func(from *jobmodel.ScheduledJob) {
			for _, key := range CacheKeyDependencies(from) {
				dependency := byKey[key]
				if dependency == nil || jobmodel.CanUseCache(dependency) || seen[key] {
					continue
				}
				seen[key] = true
				if sameProject(job, dependency) {
					visit(dependency)
					continue
				}
				mark(key)
			}
		}
		visit(job)
	}
	return needed
}

// sameProject reports whether two jobs belong to one project.
func sameProject(a, b *jobmodel.ScheduledJob) bool {
	return a.Project != nil && b.Project != nil && a.Project.ID == b.Project.ID
}
