package toolchain

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A context that is never done waits on the toolchain lock itself and takes
// it as soon as its holder releases it, whatever the poll interval; a context
// that can be done still returns its error once it is done first.
func TestLockRuntimeToolchainsWaitsOnTheMutexForABackgroundContext(t *testing.T) {
	poll := runtimeToolchainPoll
	runtimeToolchainPoll = time.Hour
	t.Cleanup(func() { runtimeToolchainPoll = poll })

	runtimeToolchainMu.Lock()
	locked := make(chan error, 1)
	go func() { locked <- lockRuntimeToolchains(context.Background()) }()
	select {
	case err := <-locked:
		t.Fatalf("lockRuntimeToolchains returned %v while the lock was held", err)
	case <-time.After(20 * time.Millisecond):
	}
	runtimeToolchainMu.Unlock()
	select {
	case err := <-locked:
		if err != nil {
			t.Fatalf("lockRuntimeToolchains = %v, want the lock", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a background context did not take the released lock: it polled instead")
	}
	runtimeToolchainMu.Unlock()

	runtimeToolchainMu.Lock()
	defer runtimeToolchainMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	canceled := make(chan error, 1)
	go func() { canceled <- lockRuntimeToolchains(ctx) }()
	cancel()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("lockRuntimeToolchains(canceled) = %v, want context.Canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a canceled context kept waiting for the lock")
	}
}
