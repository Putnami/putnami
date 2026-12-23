// Package depschange says whether a putnami command is changing the
// dependencies of a workspace: an install, a deps add, remove or prune, or an
// upgrade edits manifests first and links the packages later, and a serve that
// starts in between reads a half-installed tree.
package depschange

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"go.putnami.dev/sdk/extension/filelock"
)

// pollInterval is how often Wait asks whether the change ended.
const pollInterval = 100 * time.Millisecond

// lockPath is the lock file a dependency change holds in the workspace at
// root. It is never deleted: a waiter and a newcomer must lock one inode.
func lockPath(root string) string {
	return filepath.Join(root, ".putnami", "locks", "dependencies.lock")
}

// Hold marks the dependencies of the workspace at root as changing until
// release is called, or until the process ends. Several commands, and the
// nested ones they start, hold it together. The mark only delays a serve, so a
// lock the file system refuses leaves the command unmarked rather than failed.
//
// A workspace without a .putnami directory is not marked: no serve ran there,
// and the file would make a fresh checkout that does not ignore .putnami look
// modified to the run that installs it.
func Hold(root string) (release func()) {
	path := lockPath(root)
	if _, err := os.Stat(filepath.Join(root, ".putnami")); err != nil {
		return func() {}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return func() {}
	}
	lock, err := filelock.Acquire(path, false, false)
	if err != nil {
		return func() {}
	}
	return func() { _ = lock.Release() }
}

// Wait returns once no command changes the dependencies of the workspace at
// root, or once ctx ends. It calls waiting once, when it has to wait.
func Wait(ctx context.Context, root string, waiting func()) {
	path := lockPath(root)
	for announced := false; ; {
		if !changing(path) {
			return
		}
		if !announced {
			announced = true
			waiting()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}
	}
}

// changing reports whether a command holds the lock file at path. A missing
// file is a workspace whose dependencies no command changed yet.
func changing(path string) bool {
	if _, err := os.Stat(path); err != nil {
		return false
	}
	lock, err := filelock.Acquire(path, true, true)
	if err != nil {
		return errors.Is(err, filelock.ErrBusy)
	}
	_ = lock.Release()
	return false
}
