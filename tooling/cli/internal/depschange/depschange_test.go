package depschange

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// hangGuard bounds a wait that never ends; it never decides a pass.
const hangGuard = 10 * time.Second

func TestWaitReturnsAtOnceWhenNothingChangesTheDependencies(t *testing.T) {
	root := usedWorkspace(t)
	Wait(context.Background(), root, func() { t.Error("announced a wait with no change running") })
	Hold(root)()
	Wait(context.Background(), root, func() { t.Error("announced a wait after the change ended") })
}

func TestWaitEndsWithTheLastChange(t *testing.T) {
	root := usedWorkspace(t)
	first, second := Hold(root), Hold(root)
	waiting, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		Wait(context.Background(), root, func() { close(waiting) })
	}()
	expect(t, waiting, "the wait was never announced")
	first()
	select {
	case <-done:
		t.Fatal("the wait ended while a change still ran")
	case <-time.After(3 * pollInterval):
	}
	second()
	expect(t, done, "the wait did not end with the last change")
}

func TestWaitEndsOnCancel(t *testing.T) {
	root := usedWorkspace(t)
	defer Hold(root)()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Wait(ctx, root, cancel)
	}()
	expect(t, done, "the wait outlived its context")
}

// A fresh checkout keeps the files it was checked out with.
func TestHoldWritesNothingInAWorkspaceNoCommandUsed(t *testing.T) {
	root := t.TempDir()
	Hold(root)()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("Hold left %v (%v) in a fresh workspace", entries, err)
	}
}

// usedWorkspace is a workspace a putnami command wrote its state in.
func usedWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func expect(t *testing.T, ch <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(hangGuard):
		t.Fatal(message)
	}
}
