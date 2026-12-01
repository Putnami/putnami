package proxy

import (
	"context"
	"errors"
	"os"
	"time"

	"go.putnami.dev/sdk/extension/filelock"
)

// DropDatabases drops the kept databases of the stale record of the worktree
// whose key is key. It returns nil
// once the databases are gone, or when nothing can drop them because the
// provider's server does not run; an error keeps the record for a later
// collection.
type DropDatabases func(ctx context.Context, key string, record Record) error

// Collected is the outcome of collecting one stale record.
type Collected struct {
	Key  string
	Root string
	// Removed reports that the record was deleted.
	Removed bool
	// Err is why the record stays, nil when it was removed or found live.
	Err error
}

// Collect removes the stale records keys names, as Allocate reported them.
// It runs out of the allocation lock and within timeout (5 s when zero or
// less). For each record it waits for that worktree's lock, so a worktree
// recreated at the same root cannot run meanwhile, hands the record's kept
// databases to drop (a record that keeps databases stays when drop is nil),
// then, under the allocation lock,
// deletes the record if it is still stale and its root still absent. The
// worktree lock file stays: a lock file is never deleted while a run may
// open it.
func (w *Worktree) Collect(ctx context.Context, keys []string, timeout time.Duration, drop DropDatabases) []Collected {
	if timeout <= 0 {
		timeout = defaultCollectTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make([]Collected, 0, len(keys))
	for _, key := range keys {
		results = append(results, w.collectOne(ctx, key, drop))
	}
	return results
}

func (w *Worktree) collectOne(ctx context.Context, key string, drop DropDatabases) Collected {
	result := Collected{Key: key}
	if key == w.key {
		result.Err = errors.New("a run never collects its own record")
		return result
	}
	lock, err := acquireWaiting(ctx, w.layout.LockPath(key), w.opts.PollInterval)
	if err != nil {
		result.Err = err
		return result
	}
	defer func() { _ = lock.Release() }()

	path := w.layout.RecordPath(key)
	record, err := ReadRecord(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			result.Err = err
		}
		return result
	}
	result.Root = record.Root
	if !record.Stale || rootExists(record.Root) {
		return result
	}
	if len(record.Databases) > 0 {
		if drop == nil {
			result.Err = errors.New("the record keeps databases and nothing drops them")
			return result
		}
		if err := drop(ctx, key, record); err != nil {
			result.Err = err
			return result
		}
	}
	result.Err = w.withAllocationLock(ctx, func() error {
		current, err := ReadRecord(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !current.Stale || rootExists(current.Root) {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		result.Removed = true
		return filelock.SyncDir(w.layout.WorktreesDir())
	})
	return result
}
